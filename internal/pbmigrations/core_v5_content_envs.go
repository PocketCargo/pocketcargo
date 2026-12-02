package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		artifacts, err := txApp.FindCollectionByNameOrId("artifacts")
		if err != nil {
			return fmt.Errorf("find artifacts collection: %w", err)
		}
		kindField, ok := artifacts.Fields.GetByName("kind").(*core.SelectField)
		if !ok || kindField == nil {
			return fmt.Errorf("artifacts.kind field is missing or invalid")
		}
		kindField.Values = []string{"hook", "migration", "db"}
		if err := txApp.Save(artifacts); err != nil {
			return fmt.Errorf("save artifacts collection: %w", err)
		}

		col := core.NewBaseCollection("version_envs")
		col.Fields.Add(&core.TextField{
			Name:     "version",
			Required: true,
			Max:      100,
		})
		col.Fields.Add(&core.TextField{
			Name:     "env_key",
			Required: true,
			Max:      200,
		})
		col.Fields.Add(&core.TextField{
			Name: "env_value",
			Max:  10000,
		})
		col.Fields.Add(&core.BoolField{
			Name: "is_secret",
		})
		addTimestamps(col)

		col.AddIndex("idx_version_envs_version", false, "`version`", "")
		col.AddIndex("idx_version_envs_version_env_key", false, "`version`,`env_key`", "")
		col.AddIndex("uidx_version_envs_version_env_key", true, "`version`,`env_key`", "")

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save version_envs collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		if err := deleteCollectionIfExists(txApp, "version_envs"); err != nil {
			return fmt.Errorf("delete version_envs collection: %w", err)
		}

		artifacts, err := txApp.FindCollectionByNameOrId("artifacts")
		if err != nil {
			return fmt.Errorf("find artifacts collection: %w", err)
		}
		kindField, ok := artifacts.Fields.GetByName("kind").(*core.SelectField)
		if !ok || kindField == nil {
			return fmt.Errorf("artifacts.kind field is missing or invalid")
		}
		kindField.Values = []string{"migration"}
		if err := txApp.Save(artifacts); err != nil {
			return fmt.Errorf("save artifacts collection: %w", err)
		}
		return nil
	}, "202604160001_content_envs.go")
}
