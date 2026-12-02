package pbmigrations

import (
	"fmt"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("instances")
		if err != nil {
			return fmt.Errorf("find instances collection: %w", err)
		}

		if col.Fields.GetByName("backup_mode") == nil {
			col.Fields.Add(&core.SelectField{
				Name:      "backup_mode",
				Required:  false,
				Values:    []string{"daily_full", "streaming"},
				MaxSelect: 1,
			})
		}
		if col.Fields.GetByName("cors_origins") == nil {
			col.Fields.Add(&core.TextField{
				Name: "cors_origins",
				Max:  10000,
			})
		}
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save instances collection: %w", err)
		}

		records := []*core.Record{}
		if err := txApp.RecordQuery("instances").All(&records); err != nil {
			return fmt.Errorf("query instances records: %w", err)
		}
		for _, record := range records {
			if record == nil {
				continue
			}
			mode := strings.TrimSpace(record.GetString("backup_mode"))
			if mode == "" {
				record.Set("backup_mode", "daily_full")
				if err := txApp.Save(record); err != nil {
					return fmt.Errorf("backfill instances backup_mode: %w", err)
				}
			}
		}

		return nil
	}, func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("instances")
		if err != nil {
			return fmt.Errorf("find instances collection: %w", err)
		}

		col.Fields.RemoveByName("backup_mode")
		col.Fields.RemoveByName("cors_origins")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save instances collection: %w", err)
		}

		return nil
	}, "202604170001_instance_backup_mode_cors.go")
}
