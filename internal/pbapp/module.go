package pbapp

import (
	"context"
	"strings"

	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/authctx"
)

type Module struct{}

func NewModule() appkit.Module {
	return Module{}
}

func (Module) Name() string {
	return "pbapp"
}

func (Module) Register(builder *appkit.Builder) error {
	logger := builder.Logger().With("module", "pbapp")
	runtime := NewRuntime(builder)
	registerRuntime(builder, runtime)
	pb := pocketbase.NewWithConfig(pocketbase.Config{
		HideStartBanner: true,
		DefaultDataDir:  builder.Config().DataDir,
	})
	runtime.App = pb
	runner := newPocketBaseRunner(pb, builder.Config().HTTPAddr)
	builder.SetRunner(runner)

	pb.OnServe().Bind(&hook.Handler[*core.ServeEvent]{
		Id: "pocketcargo-core-routes",
		Func: func(e *core.ServeEvent) error {
			if err := applyServeExtensions(e, builder.Config()); err != nil {
				return err
			}
			for _, route := range builder.Routes() {
				route := route
				handler := route.Handler
				pbRoute := e.Router.Route(route.Method, route.Pattern, func(re *core.RequestEvent) error {
					req := re.Request
					if re.Auth != nil {
						req = req.WithContext(authctx.WithAuth(req.Context(), re.Auth.Id, re.Auth.Collection().Name))
					}

					handler.ServeHTTP(re.Response, req)
					return nil
				})

				switch {
				case route.AuthCollection != "":
					// Explicit binding from HandleRouteWithAuth — preferred path
					// for new edition modules (pro, cloud, ...).
					pbRoute.Bind(apis.RequireAuth(route.AuthCollection))
				case requiresUserAuth(route.Pattern):
					// Legacy hardcoded list for core routes registered via
					// HandleRoute / HandleRouteFunc.
					pbRoute.Bind(apis.RequireAuth("users"))
				}
			}
			return e.Next()
		},
	})
	builder.OnStart("pbapp", func(ctx context.Context) error {
		if err := loadMigrations(ctx, logger); err != nil {
			return err
		}
		if err := initializeAuth(ctx, logger, pb, builder); err != nil {
			return err
		}
		return startEmbeddedPocketBase(ctx, logger, runtime, pb)
	})

	builder.OnStop("pbapp", func(ctx context.Context) error {
		runtime.Ready = false
		logger.InfoContext(ctx, "PocketBase integration stopped")
		return nil
	})

	return nil
}

func requiresUserAuth(pattern string) bool {
	return hasPrefix(pattern, "/api/hosts") ||
		hasPrefix(pattern, "/api/groups") ||
		hasPrefix(pattern, "/api/instances") ||
		hasPrefix(pattern, "/api/vps") ||
		hasPrefix(pattern, "/api/settings") ||
		hasPrefix(pattern, "/api/pocketcargo/cli-auth/approve")
}

func hasPrefix(pattern string, prefix string) bool {
	return strings.HasPrefix(pattern, prefix)
}
