package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

// core_v12 wires uploaded artifacts into the generation / snapshot models:
//   - artifacts.kind gains "snapshot" (storage tarballs)
//   - db_generations and storage_snapshots gain a `source` enum value "upload"
//   - both gain a `source_artifact` field pointing back at the artifact row
//   - instances gains `current_storage_snapshot` for runtime mount resolution
//
// Conceptually: hooks/migrations are version content; db is generation content;
// storage tarballs are snapshot content. All four travel through the same
// artifact upload path (sha256-addressed, FileField storage) but link out to
// their respective lifecycle collections.
func init() {
	migrations.Register(func(txApp core.App) error {
		// artifacts.kind: add "snapshot"
		artifacts, err := txApp.FindCollectionByNameOrId("artifacts")
		if err != nil {
			return fmt.Errorf("find artifacts collection: %w", err)
		}
		artifactKind, ok := artifacts.Fields.GetByName("kind").(*core.SelectField)
		if !ok || artifactKind == nil {
			return fmt.Errorf("artifacts.kind field is missing or invalid")
		}
		artifactKind.Values = []string{"hook", "migration", "db", "snapshot"}
		if err := txApp.Save(artifacts); err != nil {
			return fmt.Errorf("save artifacts collection: %w", err)
		}

		// db_generations: extend source enum and add source_artifact
		generations, err := txApp.FindCollectionByNameOrId("db_generations")
		if err != nil {
			return fmt.Errorf("find db_generations collection: %w", err)
		}
		generationSource, ok := generations.Fields.GetByName("source").(*core.SelectField)
		if !ok || generationSource == nil {
			return fmt.Errorf("db_generations.source field is missing or invalid")
		}
		generationSource.Values = []string{"initial", "backup", "restore", "upload"}
		if generations.Fields.GetByName("source_artifact") == nil {
			generations.Fields.Add(&core.TextField{
				Name: "source_artifact",
				Max:  100,
			})
		}
		generations.AddIndex("idx_db_generations_source_artifact", false, "`source_artifact`", "`source_artifact` != ''")
		if err := txApp.Save(generations); err != nil {
			return fmt.Errorf("save db_generations collection: %w", err)
		}

		// storage_snapshots: extend source enum and add source_artifact
		snapshots, err := txApp.FindCollectionByNameOrId("storage_snapshots")
		if err != nil {
			return fmt.Errorf("find storage_snapshots collection: %w", err)
		}
		snapshotSource, ok := snapshots.Fields.GetByName("source").(*core.SelectField)
		if !ok || snapshotSource == nil {
			return fmt.Errorf("storage_snapshots.source field is missing or invalid")
		}
		snapshotSource.Values = []string{"initial", "backup", "restore", "clone", "upload"}
		if snapshots.Fields.GetByName("source_artifact") == nil {
			snapshots.Fields.Add(&core.TextField{
				Name: "source_artifact",
				Max:  100,
			})
		}
		snapshots.AddIndex("idx_storage_snapshots_source_artifact", false, "`source_artifact`", "`source_artifact` != ''")
		if err := txApp.Save(snapshots); err != nil {
			return fmt.Errorf("save storage_snapshots collection: %w", err)
		}

		// instances: add current_storage_snapshot pointer
		instances, err := txApp.FindCollectionByNameOrId("instances")
		if err != nil {
			return fmt.Errorf("find instances collection: %w", err)
		}
		if instances.Fields.GetByName("current_storage_snapshot") == nil {
			instances.Fields.Add(&core.TextField{
				Name: "current_storage_snapshot",
				Max:  255,
			})
		}
		if err := txApp.Save(instances); err != nil {
			return fmt.Errorf("save instances collection: %w", err)
		}

		return nil
	}, func(txApp core.App) error {
		instances, err := txApp.FindCollectionByNameOrId("instances")
		if err != nil {
			return fmt.Errorf("find instances collection: %w", err)
		}
		instances.Fields.RemoveByName("current_storage_snapshot")
		if err := txApp.Save(instances); err != nil {
			return fmt.Errorf("save instances collection: %w", err)
		}

		snapshots, err := txApp.FindCollectionByNameOrId("storage_snapshots")
		if err != nil {
			return fmt.Errorf("find storage_snapshots collection: %w", err)
		}
		snapshots.RemoveIndex("idx_storage_snapshots_source_artifact")
		snapshots.Fields.RemoveByName("source_artifact")
		if snapshotSource, ok := snapshots.Fields.GetByName("source").(*core.SelectField); ok && snapshotSource != nil {
			snapshotSource.Values = []string{"initial", "backup", "restore", "clone"}
		}
		if err := txApp.Save(snapshots); err != nil {
			return fmt.Errorf("save storage_snapshots collection: %w", err)
		}

		generations, err := txApp.FindCollectionByNameOrId("db_generations")
		if err != nil {
			return fmt.Errorf("find db_generations collection: %w", err)
		}
		generations.RemoveIndex("idx_db_generations_source_artifact")
		generations.Fields.RemoveByName("source_artifact")
		if generationSource, ok := generations.Fields.GetByName("source").(*core.SelectField); ok && generationSource != nil {
			generationSource.Values = []string{"initial", "backup", "restore"}
		}
		if err := txApp.Save(generations); err != nil {
			return fmt.Errorf("save db_generations collection: %w", err)
		}

		artifacts, err := txApp.FindCollectionByNameOrId("artifacts")
		if err != nil {
			return fmt.Errorf("find artifacts collection: %w", err)
		}
		if artifactKind, ok := artifacts.Fields.GetByName("kind").(*core.SelectField); ok && artifactKind != nil {
			artifactKind.Values = []string{"hook", "migration", "db"}
		}
		if err := txApp.Save(artifacts); err != nil {
			return fmt.Errorf("save artifacts collection: %w", err)
		}

		return nil
	}, "202605120001_artifact_links.go")
}
