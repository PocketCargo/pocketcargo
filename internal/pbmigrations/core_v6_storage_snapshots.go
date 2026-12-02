package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col := core.NewBaseCollection("storage_snapshots")

		col.Fields.Add(&core.TextField{
			Name:     "instance",
			Required: true,
			Max:      100,
		})
		col.Fields.Add(&core.NumberField{
			Name:     "snapshot_no",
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
			Values:    []string{"initial", "backup", "restore", "clone"},
			MaxSelect: 1,
		})
		col.Fields.Add(&core.TextField{
			Name: "storage_provider",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name:     "bucket",
			Required: true,
			Max:      255,
		})
		col.Fields.Add(&core.TextField{
			Name:     "object_prefix",
			Required: true,
			Max:      2000,
		})
		col.Fields.Add(&core.DateField{
			Name: "watermark_ts",
		})
		col.Fields.Add(&core.TextField{
			Name: "source_snapshot",
			Max:  100,
		})
		col.Fields.Add(&core.TextField{
			Name: "notes",
			Max:  2000,
		})
		col.Fields.Add(&core.JSONField{
			Name: "meta",
		})
		addTimestamps(col)

		col.AddIndex("uidx_storage_snapshots_instance_no", true, "`instance`,`snapshot_no`", "")
		col.AddIndex("idx_storage_snapshots_instance_created", false, "`instance`,`created`", "")

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save storage_snapshots collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		if err := deleteCollectionIfExists(txApp, "storage_snapshots"); err != nil {
			return fmt.Errorf("delete storage_snapshots collection: %w", err)
		}
		return nil
	}, "202604220001_core_storage_snapshots.go")
}
