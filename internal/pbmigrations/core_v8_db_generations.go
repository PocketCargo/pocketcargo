package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col := core.NewBaseCollection("db_generations")

		col.Fields.Add(&core.TextField{
			Name:     "instance",
			Required: true,
			Max:      100,
		})
		col.Fields.Add(&core.NumberField{
			Name:     "generation_no",
			Required: true,
			OnlyInt:  true,
			Min:      float64Ptr(1),
		})
		col.Fields.Add(&core.SelectField{
			Name:      "status",
			Required:  true,
			Values:    []string{"draft", "active", "superseded", "failed"},
			MaxSelect: 1,
		})
		col.Fields.Add(&core.SelectField{
			Name:      "source",
			Required:  true,
			Values:    []string{"initial", "backup", "restore"},
			MaxSelect: 1,
		})
		col.Fields.Add(&core.TextField{
			Name: "base_backup",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name: "source_generation",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name: "storage_snapshot",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name: "storage_provider",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name: "bucket",
			Max:  255,
		})
		col.Fields.Add(&core.TextField{
			Name: "object_prefix",
			Max:  2000,
		})
		col.Fields.Add(&core.TextField{
			Name: "restore_timestamp",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name: "notes",
			Max:  2000,
		})
		addTimestamps(col)

		col.AddIndex("uidx_db_generations_instance_no", true, "`instance`,`generation_no`", "")
		col.AddIndex("idx_db_generations_instance_status", false, "`instance`,`status`", "")
		col.AddIndex("idx_db_generations_base_backup", false, "`base_backup`", "`base_backup` != ''")

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save db_generations collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		if err := deleteCollectionIfExists(txApp, "db_generations"); err != nil {
			return fmt.Errorf("delete db_generations collection: %w", err)
		}
		return nil
	}, "202604240002_core_db_generations.go")
}
