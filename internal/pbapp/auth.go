package pbapp

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/appkit"
)

// initializeAuth installs the single-user enforcement hook on the PocketBase
// app. The hook short-circuits when either:
//   - the operator opted in via POCKETCARGO_CORE_ALLOW_MULTI_USER (dev backdoor)
//   - the multi_user capability is currently enabled (license-driven, set by
//     pro/cloud editions at runtime)
//
// Capability is consulted at request time so a license validator can flip it
// without restarting the server.
func initializeAuth(ctx context.Context, logger *slog.Logger, app *pocketbase.PocketBase, caps appkit.CapabilityQuery) error {
	if app == nil {
		return nil
	}

	app.OnRecordCreateRequest("users").BindFunc(func(e *core.RecordRequestEvent) error {
		if err := enforceSingleCoreUser(e.App, caps); err != nil {
			return err
		}
		return e.Next()
	})

	app.OnRecordCreateExecute("users").BindFunc(func(e *core.RecordEvent) error {
		if err := enforceSingleCoreUser(e.App, caps); err != nil {
			return err
		}
		return e.Next()
	})

	logger.InfoContext(ctx, "PocketBase auth integration enabled for core user APIs")
	return nil
}

func enforceSingleCoreUser(app core.App, caps appkit.CapabilityQuery) error {
	if multiUserAllowed(caps) {
		return nil
	}
	count, err := app.CountRecords("users")
	if err != nil {
		return err
	}
	if count > 0 {
		return apis.NewForbiddenError("this edition allows only one user account", map[string]any{
			"code": "MULTI_USER_DISABLED",
		})
	}
	return nil
}

// multiUserAllowed returns true when either the operator-controlled env var
// (dev backdoor for testing core in multi-user mode) or the capability
// (license-driven by pro/cloud) authorizes more than one user.
func multiUserAllowed(caps appkit.CapabilityQuery) bool {
	if envFlag := strings.TrimSpace(strings.ToLower(os.Getenv("POCKETCARGO_CORE_ALLOW_MULTI_USER"))); envFlag == "1" || envFlag == "true" || envFlag == "yes" || envFlag == "on" {
		return true
	}
	if caps != nil && caps.IsCapabilityEnabled("multi_user") {
		return true
	}
	return false
}
