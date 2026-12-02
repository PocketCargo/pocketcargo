package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col := core.NewBaseCollection("backups")

		col.Fields.Add(&core.TextField{
			Name:     "instance",
			Required: true,
			Max:      100,
		})
		col.Fields.Add(&core.TextField{
			Name: "task",
			Max:  100,
		})
		col.Fields.Add(&core.SelectField{
			Name:      "type",
			Required:  true,
			Values:    []string{"manual", "final_on_stop", "daily_full"},
			MaxSelect: 1,
		})
		col.Fields.Add(&core.SelectField{
			Name:      "status",
			Required:  true,
			Values:    []string{"pending", "completed", "failed"},
			MaxSelect: 1,
		})
		col.Fields.Add(&core.TextField{
			Name: "storage_path",
			Max:  2000,
		})
		col.Fields.Add(&core.NumberField{
			Name:    "file_size",
			OnlyInt: true,
			Min:     float64Ptr(0),
		})
		col.Fields.Add(&core.TextField{
			Name: "error_message",
			Max:  5000,
		})
		col.Fields.Add(&core.JSONField{
			Name: "meta",
		})
		addTimestamps(col)

		col.AddIndex("idx_backups_instance_created", false, "`instance`,`created`", "")
		col.AddIndex("idx_backups_status_created", false, "`status`,`created`", "")
		col.AddIndex("uidx_backups_task", true, "`task`", "`task` != ''")

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save backups collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		if err := deleteCollectionIfExists(txApp, "backups"); err != nil {
			return fmt.Errorf("delete backups collection: %w", err)
		}
		return nil
	}, "202604150002_core_backups.go")
}
