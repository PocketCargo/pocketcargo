package appkit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"
)

type Runner interface {
	Run(context.Context) error
}

type Builder struct {
	cfg          Config
	logger       *slog.Logger
	mux          *http.ServeMux
	routes       []RouteDef
	capsMu       sync.RWMutex
	capabilities map[string]bool
	values       map[string]any
	provMu            sync.RWMutex
	provisioners      map[string]HostProvisioner
	preBootstrapHooks []namedHostPreBootstrapHook
	preDestroyHooks   []namedHostPreDestroyHook
	startHooks   []namedStartHook
	stopHooks    []namedStopHook
	modules      []string
	runner       Runner
	hooksStarted bool
}

type App struct {
	cfg        Config
	logger     *slog.Logger
	startHooks []namedStartHook
	stopHooks  []namedStopHook
	// builder is retained so App.Capabilities() reflects runtime mutations
	// (e.g. a license validator flipping a capability post-Build). The
	// builder's capability store is shared; App does not snapshot.
	builder *Builder
	runner  Runner
}

func NewBuilder(cfg Config) *Builder {
	cfg = cfg.withDefaults()
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	builder := &Builder{
		cfg:          cfg,
		logger:       logger.With("app", cfg.AppName, "edition", cfg.Edition),
		mux:          http.NewServeMux(),
		capabilities: make(map[string]bool),
		values:       make(map[string]any),
	}
	builder.registerDefaultRoutes()
	return builder
}

func (b *Builder) Config() Config {
	return b.cfg
}

func (b *Builder) Logger() *slog.Logger {
	return b.logger
}

func (b *Builder) Handle(pattern string, handler http.Handler) {
	b.HandleRoute("", pattern, handler)
}

func (b *Builder) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	b.HandleRouteFunc("", pattern, handler)
}

func (b *Builder) HandleRoute(method string, pattern string, handler http.Handler) {
	b.handleRouteWith(method, pattern, "", handler)
}

func (b *Builder) HandleRouteFunc(method string, pattern string, handler func(http.ResponseWriter, *http.Request)) {
	b.HandleRoute(method, pattern, http.HandlerFunc(handler))
}

// HandleRouteWithAuth registers a route that the runtime (pbapp) will
// protect with PocketBase's RequireAuth middleware for the given
// collection. Use "users" for the standard user-collection token,
// "_superusers" for admin-only endpoints, or any other collection name
// the deployment defines. Pass an empty string for an unauthenticated
// route (equivalent to HandleRoute).
func (b *Builder) HandleRouteWithAuth(method string, pattern string, authCollection string, handler http.Handler) {
	b.handleRouteWith(method, pattern, authCollection, handler)
}

// HandleRouteFuncWithAuth is the http.HandlerFunc convenience form.
func (b *Builder) HandleRouteFuncWithAuth(method string, pattern string, authCollection string, handler func(http.ResponseWriter, *http.Request)) {
	b.HandleRouteWithAuth(method, pattern, authCollection, http.HandlerFunc(handler))
}

func (b *Builder) handleRouteWith(method string, pattern string, authCollection string, handler http.Handler) {
	if handler == nil {
		return
	}

	b.mux.Handle(pattern, withMethod(method, handler))
	b.routes = append(b.routes, RouteDef{
		Method:         method,
		Pattern:        pattern,
		Handler:        handler,
		AuthCollection: authCollection,
	})
}

func (b *Builder) Mux() *http.ServeMux {
	return b.mux
}

func (b *Builder) Routes() []RouteDef {
	out := make([]RouteDef, len(b.routes))
	copy(out, b.routes)
	return out
}

// RegisterCapability declares a capability with an initial value. Typically
// called at module install time by coremod / promod / cloudmod. Idempotent:
// re-registering the same name overwrites. To flip a capability after the
// app is running (e.g. from a license validator), use SetCapability.
func (b *Builder) RegisterCapability(name string, enabled bool) {
	if name == "" {
		return
	}
	b.capsMu.Lock()
	b.capabilities[name] = enabled
	b.capsMu.Unlock()
}

// SetCapability flips a capability at runtime. Safe for concurrent use.
// Intended for license validators / feature flag controllers that need to
// downgrade or upgrade capabilities while the app is serving traffic.
func (b *Builder) SetCapability(name string, enabled bool) {
	if name == "" {
		return
	}
	b.capsMu.Lock()
	b.capabilities[name] = enabled
	b.capsMu.Unlock()
}

// IsCapabilityEnabled returns the current value of a capability. Unknown
// names return false (fail-closed: an enforcement that asks "is multi_host
// enabled?" defaults to "no" when the capability isn't registered at all).
func (b *Builder) IsCapabilityEnabled(name string) bool {
	if name == "" {
		return false
	}
	b.capsMu.RLock()
	enabled, ok := b.capabilities[name]
	b.capsMu.RUnlock()
	if !ok {
		return false
	}
	return enabled
}

// Capabilities returns a point-in-time copy of all registered capabilities.
// Suitable for the /api/system/capabilities response payload; for gating
// runtime behavior, prefer IsCapabilityEnabled which reads live state.
func (b *Builder) Capabilities() CapabilitySnapshot {
	b.capsMu.RLock()
	defer b.capsMu.RUnlock()
	return CapabilitySnapshot{
		Edition:      b.cfg.Edition,
		Capabilities: copyCapabilities(b.capabilities),
	}
}

func (b *Builder) SetValue(key string, value any) {
	if key == "" {
		return
	}
	b.values[key] = value
}

func (b *Builder) Value(key string) (any, bool) {
	if key == "" {
		return nil, false
	}
	value, ok := b.values[key]
	return value, ok
}

func (b *Builder) OnStart(name string, fn StartHook) {
	if fn == nil {
		return
	}
	b.startHooks = append(b.startHooks, namedStartHook{name: name, fn: fn})
}

func (b *Builder) OnStop(name string, fn StopHook) {
	if fn == nil {
		return
	}
	b.stopHooks = append(b.stopHooks, namedStopHook{name: name, fn: fn})
}

func (b *Builder) StartHooks() []namedStartHook {
	out := make([]namedStartHook, len(b.startHooks))
	copy(out, b.startHooks)
	return out
}

func (b *Builder) StopHooks() []namedStopHook {
	out := make([]namedStopHook, len(b.stopHooks))
	copy(out, b.stopHooks)
	return out
}

func (b *Builder) RunStartHooks(ctx context.Context) error {
	for _, hook := range b.startHooks {
		if err := hook.fn(ctx); err != nil {
			return err
		}
	}
	b.hooksStarted = true
	return nil
}

func (b *Builder) RunStopHooks(ctx context.Context) error {
	if !b.hooksStarted {
		return nil
	}

	var runErr error
	for idx := len(b.stopHooks) - 1; idx >= 0; idx-- {
		hook := b.stopHooks[idx]
		if err := hook.fn(ctx); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}
	b.hooksStarted = false
	return runErr
}

func (b *Builder) Install(module Module) error {
	if module == nil {
		return nil
	}
	if err := module.Register(b); err != nil {
		return err
	}
	b.modules = append(b.modules, module.Name())
	return nil
}

func (b *Builder) SetRunner(runner Runner) {
	if runner == nil {
		return
	}
	b.runner = runner
}

func (b *Builder) Build() *App {
	runner := b.runner
	if runner == nil {
		runner = newHTTPRunner(b.cfg.HTTPAddr, b.mux)
	}

	return &App{
		cfg:        b.cfg,
		logger:     b.logger,
		startHooks: append([]namedStartHook(nil), b.startHooks...),
		stopHooks:  append([]namedStopHook(nil), b.stopHooks...),
		builder:    b,
		runner:     runner,
	}
}

func (a *App) Config() Config {
	return a.cfg
}

func (a *App) Logger() *slog.Logger {
	return a.logger
}

func (a *App) Capabilities() CapabilitySnapshot {
	if a.builder == nil {
		return CapabilitySnapshot{Edition: a.cfg.Edition, Capabilities: map[string]bool{}}
	}
	return a.builder.Capabilities()
}

// IsCapabilityEnabled forwards to the underlying builder, so post-Build
// runtime capability changes (e.g. via license validator goroutine) are
// observable from anyone holding an *App.
func (a *App) IsCapabilityEnabled(name string) bool {
	if a.builder == nil {
		return false
	}
	return a.builder.IsCapabilityEnabled(name)
}

func (a *App) Run(ctx context.Context) error {
	for _, hook := range a.startHooks {
		if err := hook.fn(ctx); err != nil {
			return err
		}
	}

	var runErr error
	if a.runner != nil {
		runErr = a.runner.Run(ctx)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()

	for idx := len(a.stopHooks) - 1; idx >= 0; idx-- {
		hook := a.stopHooks[idx]
		if err := hook.fn(shutdownCtx); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}

	return runErr
}

func (b *Builder) registerDefaultRoutes() {
	b.HandleRouteFunc(http.MethodGet, "/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"app":     b.cfg.AppName,
			"edition": b.cfg.Edition,
		})
	})

	b.HandleRouteFunc(http.MethodGet, "/api/system/capabilities", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, b.Capabilities())
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

type httpRunner struct {
	server *http.Server
}

func newHTTPRunner(addr string, handler http.Handler) Runner {
	return &httpRunner{
		server: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
		},
	}
}

func (r *httpRunner) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		if err := r.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var runErr error
	select {
	case <-ctx.Done():
	case err := <-errCh:
		runErr = err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := r.server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		runErr = errors.Join(runErr, err)
	}

	return runErr
}

func withMethod(method string, handler http.Handler) http.Handler {
	if method == "" {
		return handler
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		handler.ServeHTTP(w, r)
	})
}
