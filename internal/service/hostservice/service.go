package hostservice

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

var ErrHostStoreUnavailable = errors.New("host repository not configured")

type Service struct {
	repos store.Repositories
}

func New(repos store.Repositories) *Service {
	return &Service{repos: repos}
}

func (s *Service) GetHost(ctx context.Context, hostID string) (*domain.Host, error) {
	if s.repos.Hosts == nil {
		return nil, ErrHostStoreUnavailable
	}
	return s.repos.Hosts.GetByID(ctx, hostID)
}

func (s *Service) ListHostsByUser(ctx context.Context, userID string, limit int) ([]*domain.Host, error) {
	if s.repos.Hosts == nil {
		return nil, ErrHostStoreUnavailable
	}
	return s.repos.Hosts.ListByUser(ctx, userID, limit)
}

func (s *Service) SaveHost(ctx context.Context, host *domain.Host) error {
	if s.repos.Hosts == nil {
		return ErrHostStoreUnavailable
	}
	return s.repos.Hosts.Save(ctx, host)
}
