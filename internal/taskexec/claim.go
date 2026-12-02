package taskexec

import (
	"context"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

type TaskClaimer interface {
	ClaimPending(context.Context, string, string) (bool, error)
}

type TaskLoader interface {
	GetByID(context.Context, string) (*domain.Task, error)
}

type TaskLister interface {
	ListPendingDue(context.Context, int) ([]*domain.Task, error)
}
