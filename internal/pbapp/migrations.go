package pbapp

import (
	"context"
	"log/slog"

	"github.com/pocketcargo/pocketcargo/internal/pbmigrations"
)

func loadMigrations(ctx context.Context, logger *slog.Logger) error {
	logger.InfoContext(ctx, "core migrations registered", "count", pbmigrations.Count())
	return nil
}
