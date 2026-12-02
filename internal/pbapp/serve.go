package pbapp

import (
	"context"
	"log/slog"

	"github.com/pocketbase/pocketbase"
)

func startEmbeddedPocketBase(ctx context.Context, logger *slog.Logger, runtime *Runtime, app *pocketbase.PocketBase) error {
	runtime.Ready = true
	runtime.App = app
	logger.InfoContext(ctx, "embedded PocketBase runtime configured")
	return nil
}
