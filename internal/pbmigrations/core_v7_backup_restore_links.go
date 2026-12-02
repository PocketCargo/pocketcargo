package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		backups, err := txApp.FindCollectionByNameOrId("backups")
		if err != nil {
			return fmt.Errorf("find backups collection: %w", err)
		}

		backups.Fields.Add(&core.TextField{
			Name: "user",
			Max:  100,
		})
		backups.Fields.Add(&core.TextField{
			Name: "db_generation",
			Max:  100,
		})
		backups.Fields.Add(&core.TextField{
			Name: "storage_snapshot",
			Max:  100,
		})
		backups.AddIndex("idx_backups_user_created", false, "`user`,`created`", "`user` != ''")
		backups.AddIndex("idx_backups_storage_snapshot", false, "`storage_snapshot`", "`storage_snapshot` != ''")
		if err := txApp.Save(backups); err != nil {
			return fmt.Errorf("save backups collection: %w", err)
		}

		snapshots, err := txApp.FindCollectionByNameOrId("storage_snapshots")
		if err != nil {
			return fmt.Errorf("find storage_snapshots collection: %w", err)
		}
		snapshots.Fields.Add(&core.TextField{
			Name: "backup",
			Max:  100,
		})
		snapshots.AddIndex("idx_storage_snapshots_backup", false, "`backup`", "`backup` != ''")
		if err := txApp.Save(snapshots); err != nil {
			return fmt.Errorf("save storage_snapshots collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		backups, err := txApp.FindCollectionByNameOrId("backups")
		if err != nil {
			return fmt.Errorf("find backups collection: %w", err)
		}
		backups.Fields.RemoveByName("user")
		backups.Fields.RemoveByName("db_generation")
		backups.Fields.RemoveByName("storage_snapshot")
		backups.RemoveIndex("idx_backups_user_created")
		backups.RemoveIndex("idx_backups_storage_snapshot")
		if err := txApp.Save(backups); err != nil {
			return fmt.Errorf("save backups collection: %w", err)
		}

		snapshots, err := txApp.FindCollectionByNameOrId("storage_snapshots")
		if err != nil {
			return fmt.Errorf("find storage_snapshots collection: %w", err)
		}
		snapshots.Fields.RemoveByName("backup")
		snapshots.RemoveIndex("idx_storage_snapshots_backup")
		if err := txApp.Save(snapshots); err != nil {
			return fmt.Errorf("save storage_snapshots collection: %w", err)
		}
		return nil
	}, "202604240001_core_backup_restore_links.go")
}
