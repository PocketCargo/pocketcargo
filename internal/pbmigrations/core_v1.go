package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		if err := saveHostsCollection(txApp); err != nil {
			return fmt.Errorf("save hosts collection: %w", err)
		}
		if err := saveGroupsCollection(txApp); err != nil {
			return fmt.Errorf("save groups collection: %w", err)
		}
		if err := saveInstancesCollection(txApp); err != nil {
			return fmt.Errorf("save instances collection: %w", err)
		}
		if err := saveTasksCollection(txApp); err != nil {
			return fmt.Errorf("save tasks collection: %w", err)
		}

		return nil
	}, func(txApp core.App) error {
		for _, name := range []string{"tasks", "instances", "groups", "hosts"} {
			if err := deleteCollectionIfExists(txApp, name); err != nil {
				return fmt.Errorf("delete %s collection: %w", name, err)
			}
		}

		return nil
	}, "202604140001_core_schema.go")
}

func Count() int {
	return len(core.AppMigrations.Items())
}

func saveHostsCollection(txApp core.App) error {
	col := core.NewBaseCollection("hosts")

	col.Fields.Add(&core.TextField{
		Name:     "user",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.TextField{
		Name:     "name",
		Required: true,
		Max:      200,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "access_mode",
		Required:  true,
		Values:    []string{"local", "ssh"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.TextField{
		Name: "ip",
		Max:  255,
	})
	col.Fields.Add(&core.TextField{
		Name: "ssh_user",
		Max:  100,
	})
	col.Fields.Add(&core.NumberField{
		Name:    "ssh_port",
		OnlyInt: true,
		Min:     float64Ptr(0),
		Max:     float64Ptr(65535),
	})
	col.Fields.Add(&core.TextField{
		Name:   "ssh_key",
		Hidden: true,
		Max:    65535,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "status",
		Required:  true,
		Values:    []string{"creating", "provisioning", "running", "stopped", "deleting", "deleted", "error"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.TextField{
		Name: "error_message",
		Max:  5000,
	})
	addTimestamps(col)

	col.AddIndex("idx_hosts_user", false, "`user`", "")
	col.AddIndex("idx_hosts_status", false, "`status`", "")

	return txApp.Save(col)
}

func saveGroupsCollection(txApp core.App) error {
	col := core.NewBaseCollection("groups")

	col.Fields.Add(&core.TextField{
		Name:     "user",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.TextField{
		Name:     "host",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.TextField{
		Name:     "name",
		Required: true,
		Max:      200,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "status",
		Required:  true,
		Values:    []string{"init", "paid", "creating", "provisioning", "running", "maintenance", "deleting", "deleted", "error"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.TextField{
		Name: "error_message",
		Max:  5000,
	})
	addTimestamps(col)

	col.AddIndex("idx_groups_user", false, "`user`", "")
	col.AddIndex("idx_groups_host", false, "`host`", "")
	col.AddIndex("idx_groups_status", false, "`status`", "")
	col.AddIndex("uidx_groups_user_name", true, "`user`,`name`", "")

	return txApp.Save(col)
}

func saveInstancesCollection(txApp core.App) error {
	col := core.NewBaseCollection("instances")

	col.Fields.Add(&core.TextField{
		Name:     "group",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.TextField{
		Name:     "name",
		Required: true,
		Max:      200,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "status",
		Required:  true,
		Values:    []string{"stopped", "running", "migrating", "deleted", "error"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "retention_state",
		Required:  true,
		Values:    []string{"active", "stopped", "deleted"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.NumberField{
		Name:    "host_port",
		OnlyInt: true,
		Min:     float64Ptr(0),
		Max:     float64Ptr(65535),
	})
	col.Fields.Add(&core.TextField{
		Name: "container_id",
		Max:  255,
	})
	col.Fields.Add(&core.TextField{
		Name: "domain",
		Max:  255,
	})
	col.Fields.Add(&core.NumberField{
		Name:    "disk_limit_mb",
		OnlyInt: true,
		Min:     float64Ptr(0),
	})
	col.Fields.Add(&core.DateField{
		Name: "backup_purge_after",
	})
	col.Fields.Add(&core.DateField{
		Name: "stopped_at",
	})
	col.Fields.Add(&core.TextField{
		Name: "last_error_message",
		Max:  5000,
	})
	col.Fields.Add(&core.TextField{
		Name: "current_version_id",
		Max:  255,
	})
	col.Fields.Add(&core.TextField{
		Name: "current_generation",
		Max:  255,
	})
	addTimestamps(col)

	col.AddIndex("idx_instances_group", false, "`group`", "")
	col.AddIndex("idx_instances_status", false, "`status`", "")
	col.AddIndex("uidx_instances_group_name", true, "`group`,`name`", "")
	col.AddIndex("uidx_instances_group_host_port", true, "`group`,`host_port`", "`host_port` > 0")
	col.AddIndex("uidx_instances_domain", true, "`domain`", "`domain` != '' AND `retention_state` != 'deleted'")

	return txApp.Save(col)
}

func saveTasksCollection(txApp core.App) error {
	col := core.NewBaseCollection("tasks")

	col.Fields.Add(&core.SelectField{
		Name:      "type",
		Required:  true,
		Values:    []string{"provision_host", "start_instance", "restart_instance", "stop_instance", "destroy_instance", "purge_instance", "backup_manual", "daily_full_backup", "restore_instance_db", "sync_instance_backup_mode", "final_backup", "destroy_group", "prune_db_generation", "update_dns"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "status",
		Required:  true,
		Values:    []string{"pending", "running", "succeeded", "failed"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.TextField{
		Name: "instance",
		Max:  100,
	})
	col.Fields.Add(&core.TextField{
		Name: "group",
		Max:  100,
	})
	col.Fields.Add(&core.TextField{
		Name: "host",
		Max:  100,
	})
	col.Fields.Add(&core.TextField{
		Name: "worker_id",
		Max:  255,
	})
	col.Fields.Add(&core.JSONField{
		Name:   "payload",
		Hidden: true,
	})
	col.Fields.Add(&core.TextField{
		Name: "idempotency_key",
		Max:  255,
	})
	col.Fields.Add(&core.NumberField{
		Name:    "retry_count",
		OnlyInt: true,
		Min:     float64Ptr(0),
	})
	col.Fields.Add(&core.NumberField{
		Name:    "max_retries",
		OnlyInt: true,
		Min:     float64Ptr(0),
	})
	col.Fields.Add(&core.TextField{
		Name: "error_message",
		Max:  5000,
	})
	col.Fields.Add(&core.DateField{
		Name: "scheduled_at",
	})
	col.Fields.Add(&core.DateField{
		Name: "started_at",
	})
	col.Fields.Add(&core.DateField{
		Name: "completed_at",
	})
	addTimestamps(col)

	col.AddIndex("idx_tasks_status_scheduled_at", false, "`status`,`scheduled_at`", "")
	col.AddIndex("idx_tasks_type", false, "`type`", "")
	col.AddIndex("idx_tasks_worker_status", false, "`worker_id`,`status`", "")
	col.AddIndex("uidx_tasks_idempotency_key", true, "`idempotency_key`", "`idempotency_key` != ''")

	return txApp.Save(col)
}

func addTimestamps(col *core.Collection) {
	col.Fields.Add(&core.AutodateField{
		Name:     "created",
		OnCreate: true,
	})
	col.Fields.Add(&core.AutodateField{
		Name:     "updated",
		OnCreate: true,
		OnUpdate: true,
	})
}

func deleteCollectionIfExists(app core.App, name string) error {
	col, err := app.FindCollectionByNameOrId(name)
	if err != nil || col == nil {
		return nil
	}

	return app.Delete(col)
}

func float64Ptr(value float64) *float64 {
	return &value
}
