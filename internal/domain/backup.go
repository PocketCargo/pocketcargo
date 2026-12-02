package domain

import "time"

type BackupType string

const (
	BackupTypeManual      BackupType = "manual"
	BackupTypeFinalOnStop BackupType = "final_on_stop"
	BackupTypeDailyFull   BackupType = "daily_full"
)

// IsRestorableBackup reports whether the backup type contains a complete
// database snapshot that can be restored through the product API.
func (t BackupType) IsRestorableBackup() bool {
	switch t {
	case BackupTypeManual, BackupTypeFinalOnStop, BackupTypeDailyFull:
		return true
	default:
		return false
	}
}

type BackupStatus string

const (
	BackupStatusPending   BackupStatus = "pending"
	BackupStatusCompleted BackupStatus = "completed"
	BackupStatusFailed    BackupStatus = "failed"
)

type Backup struct {
	ID                string
	UserID            string
	InstanceID        string
	TaskID            string
	Type              BackupType
	Status            BackupStatus
	DBGeneration      string
	StorageSnapshotID string
	StoragePath       string
	FileSize          int64
	ErrorMessage      string
	Meta              map[string]any
	CreatedAt         time.Time
	UpdatedAt         time.Time
}
