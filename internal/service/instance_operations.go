package service

import (
	"github.com/pocketbase/dbx"
	pbcore "github.com/pocketbase/pocketbase/core"
)

// InstanceOperationBusy must be checked in the same transaction as reservation.
func InstanceOperationBusy(app pbcore.App, instanceID string) (bool, error) {
	rows, err := app.FindRecordsByFilter("tasks", "instance={:instance} && (type='publish_version' || type='start_instance' || type='restart_instance' || type='stop_instance' || type='destroy_instance' || type='purge_instance' || type='restore_instance_db' || type='backup_manual' || type='daily_full_backup' || type='final_backup') && (status='pending' || status='running')", "", 1, 0, dbx.Params{"instance": instanceID})
	return len(rows) > 0, err
}
