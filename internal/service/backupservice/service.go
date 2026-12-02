package backupservice

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/store"
)

var ErrBackupStoreUnavailable = errors.New("backup repository not configured")

type Service struct {
	repos store.Repositories
}

func New(repos store.Repositories) *Service {
	return &Service{repos: repos}
}

func (s *Service) GetBackup(ctx context.Context, backupID string) (*domain.Backup, error) {
	if s.repos.Backups == nil {
		return nil, ErrBackupStoreUnavailable
	}
	return s.repos.Backups.GetByID(ctx, backupID)
}

func (s *Service) GetBackupByTaskID(ctx context.Context, taskID string) (*domain.Backup, error) {
	if s.repos.Backups == nil {
		return nil, ErrBackupStoreUnavailable
	}
	return s.repos.Backups.GetByTaskID(ctx, taskID)
}

func (s *Service) ListBackupsByInstance(ctx context.Context, instanceID string, limit int) ([]*domain.Backup, error) {
	if s.repos.Backups == nil {
		return nil, ErrBackupStoreUnavailable
	}
	return s.repos.Backups.ListByInstance(ctx, instanceID, limit)
}

func (s *Service) DeleteBackup(ctx context.Context, backupID string) error {
	if s.repos.Backups == nil {
		return ErrBackupStoreUnavailable
	}
	return s.repos.Backups.Delete(ctx, backupID)
}

func (s *Service) SaveBackup(ctx context.Context, backup *domain.Backup) error {
	if s.repos.Backups == nil {
		return ErrBackupStoreUnavailable
	}
	return s.repos.Backups.Save(ctx, backup)
}
