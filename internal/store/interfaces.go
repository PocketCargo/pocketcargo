package store

import (
	"context"
	"errors"

	"github.com/pocketcargo/pocketcargo/internal/domain"
)

var ErrNotImplemented = errors.New("store implementation not provided")

type HostRepository interface {
	GetByID(context.Context, string) (*domain.Host, error)
	ListByUser(context.Context, string, int) ([]*domain.Host, error)
	Save(context.Context, *domain.Host) error
}

type GroupRepository interface {
	GetByID(context.Context, string) (*domain.Group, error)
	ListByUser(context.Context, string, int) ([]*domain.Group, error)
	Save(context.Context, *domain.Group) error
}

type InstanceRepository interface {
	GetByID(context.Context, string) (*domain.Instance, error)
	ListByGroup(context.Context, string, int) ([]*domain.Instance, error)
	ListActiveByGroup(context.Context, string, int) ([]*domain.Instance, error)
	Delete(context.Context, string) error
	Save(context.Context, *domain.Instance) error
}

type TaskFilter struct {
	UserID     string
	Status     domain.TaskStatus
	Type       domain.TaskType
	InstanceID string
	GroupID    string
	HostID     string
	Limit      int
}

type TaskRepository interface {
	GetByID(context.Context, string) (*domain.Task, error)
	Save(context.Context, *domain.Task) error
	ClaimPending(context.Context, string, string) (bool, error)
	ListPendingDue(context.Context, int) ([]*domain.Task, error)
	List(context.Context, TaskFilter) ([]*domain.Task, error)
}

type BackupRepository interface {
	GetByID(context.Context, string) (*domain.Backup, error)
	GetByTaskID(context.Context, string) (*domain.Backup, error)
	ListByInstance(context.Context, string, int) ([]*domain.Backup, error)
	Delete(context.Context, string) error
	Save(context.Context, *domain.Backup) error
}

type Repositories struct {
	Hosts     HostRepository
	Groups    GroupRepository
	Instances InstanceRepository
	Tasks     TaskRepository
	Backups   BackupRepository
}
