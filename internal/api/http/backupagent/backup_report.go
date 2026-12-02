package backupagentapi

import (
	"context"
	"database/sql"
	"errors"

	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/service"
	"github.com/pocketcargo/pocketcargo/internal/store/pbstore"
)

// A request report updates only the row allocated by its controller operation.
// Cron reports continue creating independent daily-full rows.
func saveBackupReport(ctx context.Context, services service.Services, report *domain.Backup, backupID, taskID string) (*domain.Backup, error) {
	if backupID == "" {
		if taskID != "" {
			return nil, errors.New("task report requires backup_id")
		}
		return report, services.Backups.SaveBackup(ctx, report)
	}
	var saved *domain.Backup
	err := services.App.RunInTransaction(func(tx pbcore.App) error {
		scoped := service.NewServices(pbstore.NewRepositories(tx), tx)
		existing, err := scoped.Backups.GetBackup(ctx, backupID)
		if err != nil {
			return err
		}
		if existing.InstanceID != report.InstanceID || existing.UserID != report.UserID || existing.Type != report.Type || existing.TaskID != taskID || existing.DBGeneration != report.DBGeneration {
			return errors.New("backup report identity mismatch")
		}
		if existing.Status == domain.BackupStatusCompleted {
			if report.Status != domain.BackupStatusCompleted || report.StoragePath != existing.StoragePath {
				return errors.New("completed backup cannot be replaced")
			}
			saved = existing
			return nil
		}
		existing.Status = report.Status
		existing.StoragePath = report.StoragePath
		existing.FileSize = report.FileSize
		existing.ErrorMessage = report.ErrorMessage
		existing.Meta = report.Meta
		if err = scoped.Backups.SaveBackup(ctx, existing); err != nil {
			return err
		}
		saved = existing
		return nil
	})
	return saved, err
}

func backupTaskInProgress(ctx context.Context, services service.Services, backup *domain.Backup) (bool, error) {
	if backup.TaskID == "" {
		return false, nil
	}
	task, err := services.Tasks.GetTask(ctx, backup.TaskID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return task.Status == domain.TaskStatusPending || task.Status == domain.TaskStatusRunning, nil
}
