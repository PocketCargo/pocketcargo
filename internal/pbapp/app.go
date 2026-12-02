package pbapp

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
)

type Runtime struct {
	Ready bool
	App   *pocketbase.PocketBase
}

func NewRuntime(_ *appkit.Builder) *Runtime {
	return &Runtime{}
}

type pocketBaseRunner struct {
	app      *pocketbase.PocketBase
	httpAddr string
}

func newPocketBaseRunner(app *pocketbase.PocketBase, httpAddr string) appkit.Runner {
	return &pocketBaseRunner{
		app:      app,
		httpAddr: httpAddr,
	}
}

func (r *pocketBaseRunner) Run(ctx context.Context) error {
	if r.app == nil {
		return errors.New("pocketbase app is nil")
	}
	if !r.app.IsBootstrapped() {
		if err := r.app.Bootstrap(); err != nil {
			return err
		}
	}

	httpAddr := normalizeHTTPAddr(r.httpAddr)
	errCh := make(chan error, 1)

	go func() {
		errCh <- apis.Serve(r.app, apis.ServeConfig{
			HttpAddr:        httpAddr,
			ShowStartBanner: false,
			AllowedOrigins:  []string{"*"},
		})
	}()

	select {
	case <-ctx.Done():
		_ = r.app.OnTerminate().Trigger(&core.TerminateEvent{App: r.app}, func(e *core.TerminateEvent) error {
			return e.App.ResetBootstrapState()
		})
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func normalizeHTTPAddr(addr string) string {
	if addr == "" {
		return "0.0.0.0:8090"
	}
	if strings.HasPrefix(addr, ":") {
		return "0.0.0.0" + addr
	}
	return addr
}
