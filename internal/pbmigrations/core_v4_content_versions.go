package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		if err := saveInstanceVersionsCollection(txApp); err != nil {
			return fmt.Errorf("save instance_versions collection: %w", err)
		}
		if err := saveArtifactsCollection(txApp); err != nil {
			return fmt.Errorf("save artifacts collection: %w", err)
		}
		if err := saveVersionArtifactsCollection(txApp); err != nil {
			return fmt.Errorf("save version_artifacts collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		for _, name := range []string{"version_artifacts", "artifacts", "instance_versions"} {
			if err := deleteCollectionIfExists(txApp, name); err != nil {
				return fmt.Errorf("delete %s collection: %w", name, err)
			}
		}
		return nil
	}, "202604150003_core_content_versions.go")
}

func saveInstanceVersionsCollection(txApp core.App) error {
	col := core.NewBaseCollection("instance_versions")

	col.Fields.Add(&core.TextField{
		Name:     "instance",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.NumberField{
		Name:     "version_no",
		Required: true,
		OnlyInt:  true,
		Min:      float64Ptr(1),
	})
	col.Fields.Add(&core.SelectField{
		Name:      "status",
		Required:  true,
		Values:    []string{"draft", "active", "archived"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.TextField{
		Name: "source",
		Max:  100,
	})
	addTimestamps(col)

	col.AddIndex("idx_instance_versions_instance_status", false, "`instance`,`status`", "")
	col.AddIndex("idx_instance_versions_instance_version_no", false, "`instance`,`version_no`", "")
	col.AddIndex("uidx_instance_versions_instance_version_no", true, "`instance`,`version_no`", "")
	col.AddIndex("uidx_instance_versions_instance_draft", true, "`instance`,`status`", "`status` = 'draft'")
	col.AddIndex("uidx_instance_versions_instance_active", true, "`instance`,`status`", "`status` = 'active'")

	return txApp.Save(col)
}

func saveArtifactsCollection(txApp core.App) error {
	col := core.NewBaseCollection("artifacts")

	col.Fields.Add(&core.TextField{
		Name:     "instance",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.SelectField{
		Name:      "kind",
		Required:  true,
		Values:    []string{"migration"},
		MaxSelect: 1,
	})
	col.Fields.Add(&core.TextField{
		Name:     "path",
		Required: true,
		Max:      1000,
	})
	col.Fields.Add(&core.FileField{
		Name:      "file",
		Required:  true,
		MaxSelect: 1,
		MaxSize:   5 << 20,
	})
	col.Fields.Add(&core.TextField{
		Name:     "sha256",
		Required: true,
		Max:      128,
	})
	col.Fields.Add(&core.NumberField{
		Name:     "size",
		Required: true,
		OnlyInt:  true,
		Min:      float64Ptr(0),
	})
	col.Fields.Add(&core.BoolField{
		Name: "is_deleted",
	})
	addTimestamps(col)

	col.AddIndex("idx_artifacts_instance_kind_created", false, "`instance`,`kind`,`created`", "")
	col.AddIndex("idx_artifacts_instance_sha256", false, "`instance`,`sha256`", "")
	col.AddIndex("idx_artifacts_instance_path", false, "`instance`,`path`", "")

	return txApp.Save(col)
}

func saveVersionArtifactsCollection(txApp core.App) error {
	col := core.NewBaseCollection("version_artifacts")

	col.Fields.Add(&core.TextField{
		Name:     "version",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.TextField{
		Name:     "artifact",
		Required: true,
		Max:      100,
	})
	col.Fields.Add(&core.TextField{
		Name:     "target_path",
		Required: true,
		Max:      1000,
	})
	addTimestamps(col)

	col.AddIndex("idx_version_artifacts_version", false, "`version`", "")
	col.AddIndex("idx_version_artifacts_artifact", false, "`artifact`", "")
	col.AddIndex("uidx_version_artifacts_version_target_path", true, "`version`,`target_path`", "")

	return txApp.Save(col)
}
