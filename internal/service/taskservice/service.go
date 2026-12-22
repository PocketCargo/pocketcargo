package taskservice

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

var ErrTaskStoreUnavailable = errors.New("task repository not configured")

type Service struct {
	repos store.Repositories
}

func New(repos store.Repositories) *Service {
	return &Service{repos: repos}
}

func (s *Service) GetTask(ctx context.Context, taskID string) (*domain.Task, error) {
	if s.repos.Tasks == nil {
		return nil, ErrTaskStoreUnavailable
	}
	return s.repos.Tasks.GetByID(ctx, taskID)
}

func (s *Service) SaveTask(ctx context.Context, task *domain.Task) error {
	if s.repos.Tasks == nil {
		return ErrTaskStoreUnavailable
	}
	return s.repos.Tasks.Save(ctx, task)
}

func (s *Service) ClaimPendingTask(ctx context.Context, taskID string, workerID string) (bool, error) {
	if s.repos.Tasks == nil {
		return false, ErrTaskStoreUnavailable
	}
	return s.repos.Tasks.ClaimPending(ctx, taskID, workerID)
}

func (s *Service) ListPendingDueTasks(ctx context.Context, limit int) ([]*domain.Task, error) {
	if s.repos.Tasks == nil {
		return nil, ErrTaskStoreUnavailable
	}
	return s.repos.Tasks.ListPendingDue(ctx, limit)
}

func (s *Service) ListTasks(ctx context.Context, filter store.TaskFilter) ([]*domain.Task, error) {
	if s.repos.Tasks == nil {
		return nil, ErrTaskStoreUnavailable
	}
	return s.repos.Tasks.List(ctx, filter)
}
