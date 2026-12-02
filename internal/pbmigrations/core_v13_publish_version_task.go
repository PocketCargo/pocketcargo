package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

// core_v13 adds "publish_version" to the tasks.type enum. Publish HTTP handlers
// now queue this task instead of directly queueing restart/start; the new task
// is responsible for synchronizing artifact files to the host filesystem (per-
// version / per-generation / per-snapshot directories) before chaining the
// runtime action.
func init() {
	migrations.Register(func(txApp core.App) error {
		tasks, err := txApp.FindCollectionByNameOrId("tasks")
		if err != nil {
			return fmt.Errorf("find tasks collection: %w", err)
		}
		typeField, ok := tasks.Fields.GetByName("type").(*core.SelectField)
		if !ok || typeField == nil {
			return fmt.Errorf("tasks.type field is missing or invalid")
		}
		typeField.Values = []string{
			"provision_host",
			"start_instance",
			"restart_instance",
			"stop_instance",
			"destroy_instance",
			"purge_instance",
			"backup_manual",
			"daily_full_backup",
			"restore_instance_db",
			"sync_instance_backup_mode",
			"final_backup",
			"destroy_group",
			"prune_db_generation",
			"update_dns",
			"publish_version",
		}
		if err := txApp.Save(tasks); err != nil {
			return fmt.Errorf("save tasks collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		tasks, err := txApp.FindCollectionByNameOrId("tasks")
		if err != nil {
			return fmt.Errorf("find tasks collection: %w", err)
		}
		if typeField, ok := tasks.Fields.GetByName("type").(*core.SelectField); ok && typeField != nil {
			typeField.Values = []string{
				"provision_host",
				"start_instance",
				"restart_instance",
				"stop_instance",
				"destroy_instance",
				"purge_instance",
				"backup_manual",
				"daily_full_backup",
				"restore_instance_db",
				"sync_instance_backup_mode",
				"final_backup",
				"destroy_group",
				"prune_db_generation",
				"update_dns",
			}
		}
		if err := txApp.Save(tasks); err != nil {
			return fmt.Errorf("save tasks collection: %w", err)
		}
		return nil
	}, "202605120002_publish_version_task.go")
}
