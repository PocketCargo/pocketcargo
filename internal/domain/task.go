package domain

import "time"

type TaskStatus string

const (
	TaskStatusPending   TaskStatus = "pending"
	TaskStatusRunning   TaskStatus = "running"
	TaskStatusSucceeded TaskStatus = "succeeded"
	TaskStatusFailed    TaskStatus = "failed"
)

type TaskType string

const (
	TaskTypeProvisionHost     TaskType = "provision_host"
	TaskTypeStartInstance     TaskType = "start_instance"
	TaskTypeRestartInstance   TaskType = "restart_instance"
	TaskTypeStopInstance      TaskType = "stop_instance"
	TaskTypeDestroyInstance   TaskType = "destroy_instance"
	TaskTypePurgeInstance     TaskType = "purge_instance"
	TaskTypeBackupManual      TaskType = "backup_manual"
	TaskTypeDailyFullBackup   TaskType = "daily_full_backup"
	TaskTypeRestoreInstanceDB TaskType = "restore_instance_db"
	TaskTypeSyncBackupMode    TaskType = "sync_instance_backup_mode"
	TaskTypeFinalBackup       TaskType = "final_backup"
	TaskTypeDestroyGroup      TaskType = "destroy_group"
	TaskTypePruneDBGeneration TaskType = "prune_db_generation"
	TaskTypeUpdateDNS         TaskType = "update_dns"
	TaskTypePublishVersion    TaskType = "publish_version"
	TaskTypePruneOldVersions  TaskType = "prune_old_versions"
	TaskTypeUpgradeAgent      TaskType = "upgrade_agent"
)

type Task struct {
	ID             string
	Type           TaskType
	Status         TaskStatus
	InstanceID     string
	GroupID        string
	HostID         string
	WorkerID       string
	Payload        map[string]any
	IdempotencyKey string
	RetryCount     int
	MaxRetries     int
	ErrorMessage   string
	ScheduledAt    *time.Time
	StartedAt      *time.Time
	CompletedAt    *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (t TaskType) Valid() bool {
	switch t {
	case TaskTypeProvisionHost, TaskTypeStartInstance, TaskTypeRestartInstance, TaskTypeStopInstance,
		TaskTypeDestroyInstance, TaskTypePurgeInstance, TaskTypeBackupManual, TaskTypeDailyFullBackup,
		TaskTypeRestoreInstanceDB, TaskTypeSyncBackupMode, TaskTypeFinalBackup, TaskTypeDestroyGroup,
		TaskTypePruneDBGeneration, TaskTypeUpdateDNS, TaskTypePublishVersion, TaskTypePruneOldVersions,
		TaskTypeUpgradeAgent:
		return true
	default:
		return false
	}
}

func (s TaskStatus) Valid() bool {
	switch s {
	case TaskStatusPending, TaskStatusRunning, TaskStatusSucceeded, TaskStatusFailed:
		return true
	default:
		return false
	}
}
