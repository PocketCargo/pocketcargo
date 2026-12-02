package groupservice

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

var ErrGroupStoreUnavailable = errors.New("group repository not configured")

type Service struct {
	repos store.Repositories
}

func New(repos store.Repositories) *Service {
	return &Service{repos: repos}
}

func (s *Service) GetGroup(ctx context.Context, groupID string) (*domain.Group, error) {
	if s.repos.Groups == nil {
		return nil, ErrGroupStoreUnavailable
	}
	return s.repos.Groups.GetByID(ctx, groupID)
}

func (s *Service) ListGroupsByUser(ctx context.Context, userID string, limit int) ([]*domain.Group, error) {
	if s.repos.Groups == nil {
		return nil, ErrGroupStoreUnavailable
	}
	return s.repos.Groups.ListByUser(ctx, userID, limit)
}

func (s *Service) SaveGroup(ctx context.Context, group *domain.Group) error {
	if s.repos.Groups == nil {
		return ErrGroupStoreUnavailable
	}
	return s.repos.Groups.Save(ctx, group)
}
