package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

// core_v14 adds paired_generation and paired_storage_snapshot to
// instance_versions. When a version is promoted to active (publish), the
// publish handler records which db_generations.id and storage_snapshots.id
// were active alongside it. This lets a rollback API restore all three
// pointers (current_version_id / current_generation / current_storage_snapshot)
// in lockstep, so the rolled-back container's mounts match what it had at
// original publish time.
//
// These fields are nullable (text). For pre-v14 published versions the
// fields are empty and rollback falls back to using whatever generation /
// snapshot were active when the rollback is invoked.
func init() {
	migrations.Register(func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("instance_versions")
		if err != nil {
			return fmt.Errorf("find instance_versions collection: %w", err)
		}
		if col.Fields.GetByName("paired_generation") == nil {
			col.Fields.Add(&core.TextField{
				Name: "paired_generation",
				Max:  100,
			})
		}
		if col.Fields.GetByName("paired_storage_snapshot") == nil {
			col.Fields.Add(&core.TextField{
				Name: "paired_storage_snapshot",
				Max:  100,
			})
		}
		col.AddIndex("idx_instance_versions_paired_generation", false, "`paired_generation`", "`paired_generation` != ''")
		col.AddIndex("idx_instance_versions_paired_storage_snapshot", false, "`paired_storage_snapshot`", "`paired_storage_snapshot` != ''")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save instance_versions collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("instance_versions")
		if err != nil {
			return fmt.Errorf("find instance_versions collection: %w", err)
		}
		col.RemoveIndex("idx_instance_versions_paired_generation")
		col.RemoveIndex("idx_instance_versions_paired_storage_snapshot")
		col.Fields.RemoveByName("paired_generation")
		col.Fields.RemoveByName("paired_storage_snapshot")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save instance_versions collection: %w", err)
		}
		return nil
	}, "202605120003_version_pairing.go")
}
