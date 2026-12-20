package instanceservice

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

var ErrInstanceStoreUnavailable = errors.New("instance repository not configured")

type Service struct {
	repos store.Repositories
}

func New(repos store.Repositories) *Service {
	return &Service{repos: repos}
}

func (s *Service) GetInstance(ctx context.Context, instanceID string) (*domain.Instance, error) {
	if s.repos.Instances == nil {
		return nil, ErrInstanceStoreUnavailable
	}
	return s.repos.Instances.GetByID(ctx, instanceID)
}

func (s *Service) ListInstancesByGroup(ctx context.Context, groupID string, limit int) ([]*domain.Instance, error) {
	if s.repos.Instances == nil {
		return nil, ErrInstanceStoreUnavailable
	}
	return s.repos.Instances.ListByGroup(ctx, groupID, limit)
}

func (s *Service) ListActiveInstancesByGroup(ctx context.Context, groupID string, limit int) ([]*domain.Instance, error) {
	if s.repos.Instances == nil {
		return nil, ErrInstanceStoreUnavailable
	}
	return s.repos.Instances.ListActiveByGroup(ctx, groupID, limit)
}

func (s *Service) SaveInstance(ctx context.Context, instance *domain.Instance) error {
	if s.repos.Instances == nil {
		return ErrInstanceStoreUnavailable
	}
	return s.repos.Instances.Save(ctx, instance)
}

func (s *Service) DeleteInstance(ctx context.Context, instanceID string) error {
	if s.repos.Instances == nil {
		return ErrInstanceStoreUnavailable
	}
	return s.repos.Instances.Delete(ctx, instanceID)
}
